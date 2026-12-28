// The Review tab: the suggestions and the translations waiting for the person
// across projects. A language opens its collections, and a collection opens
// its deck over the tabs. In a wide window the list stays on the left, beside
// the texts of a suggestion or the collections of a language.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { offlineLayout } from "../../../components/OfflineLine";
import { useWide } from "../../../components/Pane";
import { SplitLayout, useDetailOptions } from "../../../components/SplitLayout";
import { tabRoot, useStackOptions } from "../../../components/stackOptions";
import { SuggestionChoice } from "../../../lib/suggestionChoice";
import Review from "./index";

export const unstable_settings = { anchor: "index" };

export default function ReviewLayout() {
  const wide = useWide();
  const options = { ...useStackOptions(), ...useDetailOptions() };
  // A header with a colour has its own room, so the bar over the texts of a
  // suggestion is below it.
  const page = String(useCSSVariable("--color-background"));
  const beside = { title: "", headerStyle: { backgroundColor: page }, headerShadowVisible: false };
  return (
    <SuggestionChoice>
      <SplitLayout tab="review" list={<Review />}>
        <Stack screenOptions={options} screenLayout={offlineLayout}>
          <Stack.Screen name="index" options={wide ? beside : { ...tabRoot, title: t("Review") }} />
          <Stack.Screen name="[ws]/[project]/[locale]" options={{ title: t("Collections") }} />
        </Stack>
      </SplitLayout>
    </SuggestionChoice>
  );
}
